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
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
)

// authRecorder is a fake OTLP collector that records each export's authorization header.
type authRecorder struct {
	coltracepb.UnimplementedTraceServiceServer
	mu   sync.Mutex
	auth []string
}

func (r *authRecorder) Export(ctx context.Context, _ *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	r.mu.Lock()
	r.auth = append(r.auth, strings.Join(md.Get("authorization"), ","))
	r.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func (r *authRecorder) headers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.auth...)
}

// startAuthRecorder serves the fake collector, over TLS when creds is not nil, and returns its address.
func startAuthRecorder(t *testing.T, creds credentials.TransportCredentials) (*authRecorder, string) {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var opts []grpc.ServerOption
	if creds != nil {
		opts = append(opts, grpc.Creds(creds))
	}
	srv := grpc.NewServer(opts...)
	rec := &authRecorder{}
	coltracepb.RegisterTraceServiceServer(srv, rec)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return rec, lis.Addr().String()
}

// newTestCA returns a CA certificate PEM and a server certificate for 127.0.0.1 signed by it.
func newTestCA(t *testing.T) ([]byte, tls.Certificate) {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test collector CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	require.NoError(t, err)
	caCert, err := x509.ParseCertificate(caDER)
	require.NoError(t, err)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "otel-collector"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	require.NoError(t, err)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}),
		tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	return path
}

// exportOnce sends one span straight through an exporter built from exporterOptions, without retries.
func exportOnce(t *testing.T, tc config.TracingConfig, addr string, token *WorkloadToken) error {
	t.Helper()
	opts, err := exporterOptions(tc, addr, token)
	require.NoError(t, err)
	opts = append(opts, otlptracegrpc.WithRetry(otlptracegrpc.RetryConfig{Enabled: false}))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	exp, err := otlptracegrpc.New(ctx, opts...)
	require.NoError(t, err)
	defer func() { _ = exp.Shutdown(context.Background()) }()
	return exp.ExportSpans(ctx, tracetest.SpanStubs{{Name: "span"}}.Snapshots())
}

func captureLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestWorkloadToken_HeaderUsesNewestToken(t *testing.T) {
	w := NewWorkloadToken()
	w.Set("token-1", time.Now().Add(15*time.Minute))
	w.Set("token-2", time.Now().Add(15*time.Minute))

	md, err := w.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"authorization": "Bearer token-2"}, md)
}

func TestWorkloadToken_NoHeaderWithoutValidToken(t *testing.T) {
	now := time.Now()
	w := NewWorkloadToken()
	w.now = func() time.Time { return now }

	md, err := w.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.Empty(t, md, "no token yet")

	w.Set("token-1", now.Add(time.Minute))
	w.now = func() time.Time { return now.Add(time.Minute) }
	md, err = w.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.Empty(t, md, "expired token")

	w.Set("token-2", now.Add(15*time.Minute))
	w.Clear()
	md, err = w.GetRequestMetadata(context.Background())
	require.NoError(t, err)
	assert.Empty(t, md, "cleared token")
}

func TestWorkloadToken_LogsOncePerStateChangeAndNeverTheToken(t *testing.T) {
	logs := captureLogs(t)
	now := time.Now()
	w := NewWorkloadToken()
	w.now = func() time.Time { return now }
	export := func() {
		_, err := w.GetRequestMetadata(context.Background())
		require.NoError(t, err)
	}

	export()
	export()
	w.Set("secret-token-1", now.Add(time.Minute))
	export()
	export()
	w.Set("secret-token-2", now.Add(time.Minute))
	export()
	w.now = func() time.Time { return now.Add(2 * time.Minute) }
	export()
	export()

	out := logs.String()
	assert.Equal(t, 1, strings.Count(out, "none received from gateway-controller"))
	assert.Equal(t, 1, strings.Count(out, "Exporting spans with the workload token"))
	assert.Equal(t, 1, strings.Count(out, "the newest one expired"))
	assert.NotContains(t, out, "secret-token")
}

func TestWorkloadToken_AllowsPlaintextAndRedactsString(t *testing.T) {
	w := NewWorkloadToken()
	w.Set("secret-token", time.Now().Add(time.Minute))
	assert.False(t, w.RequireTransportSecurity())
	assert.NotContains(t, fmt.Sprint(w), "secret-token")
	assert.NotContains(t, fmt.Sprintf("%v %s %+v", w, w, w), "secret-token")
}

func TestExporterOptions_VerifiesCollectorAgainstRootCA(t *testing.T) {
	caPEM, serverCert := newTestCA(t)
	otherCAPEM, _ := newTestCA(t)
	rec, addr := startAuthRecorder(t, credentials.NewTLS(&tls.Config{
		Certificates: []tls.Certificate{serverCert},
		MinVersion:   tls.VersionTLS12,
	}))
	token := NewWorkloadToken()
	token.Set("tls-token", time.Now().Add(15*time.Minute))

	trusted := config.TracingConfig{RootCAFile: writeFile(t, caPEM)}
	require.NoError(t, exportOnce(t, trusted, addr, token))
	assert.Equal(t, []string{"Bearer tls-token"}, rec.headers())

	untrusted := config.TracingConfig{RootCAFile: writeFile(t, otherCAPEM)}
	require.Error(t, exportOnce(t, untrusted, addr, token))
	assert.Len(t, rec.headers(), 1, "an unverified collector never receives the token")
}

func TestExporterOptions_RejectsUnusableRootCA(t *testing.T) {
	_, err := exporterOptions(config.TracingConfig{RootCAFile: filepath.Join(t.TempDir(), "missing.pem")}, "collector:4317", nil)
	require.Error(t, err)

	_, err = exporterOptions(config.TracingConfig{RootCAFile: writeFile(t, []byte("not a certificate"))}, "collector:4317", nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no PEM certificate")
}

func TestExporterOptions_NoTokenSendsNoHeader(t *testing.T) {
	rec, addr := startAuthRecorder(t, nil)
	require.NoError(t, exportOnce(t, config.TracingConfig{Insecure: true}, addr, nil))
	assert.Equal(t, []string{""}, rec.headers())
}

// TestInitTracer_SendsWorkloadTokenAcrossTokenChange exports over plaintext, as on a private network.
func TestInitTracer_SendsWorkloadTokenAcrossTokenChange(t *testing.T) {
	rec, addr := startAuthRecorder(t, nil)
	token := NewWorkloadToken()
	shutdown, err := InitTracer(&config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           addr,
			Insecure:           true,
			SendWorkloadToken:  true,
			BatchTimeout:       time.Hour,
			MaxExportBatchSize: 512,
			SamplingRate:       1.0,
		},
	}, token)
	require.NoError(t, err)
	t.Cleanup(shutdown)

	tp, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider)
	require.True(t, ok)
	export := func() {
		_, span := tp.Tracer("test").Start(context.Background(), "request")
		span.End()
		require.NoError(t, tp.ForceFlush(context.Background()))
	}

	export()
	token.Set("token-1", time.Now().Add(15*time.Minute))
	export()
	token.Set("token-2", time.Now().Add(15*time.Minute))
	export()
	token.Set("token-3", time.Now().Add(-time.Second))
	export()

	assert.Equal(t, []string{"", "Bearer token-1", "Bearer token-2", ""}, rec.headers())
}
