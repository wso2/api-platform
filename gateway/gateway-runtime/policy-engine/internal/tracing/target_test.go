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
	"log/slog"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
)

// fakeExporter counts the spans it exports and whether it was shut down; with block set an
// export waits for it to close.
type fakeExporter struct {
	block    chan struct{}
	started  chan struct{}
	spans    atomic.Int64
	shutdown atomic.Bool
}

func (f *fakeExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	if f.started != nil {
		select {
		case f.started <- struct{}{}:
		default:
		}
	}
	if f.block != nil {
		<-f.block
	}
	f.spans.Add(int64(len(spans)))
	return nil
}

func (f *fakeExporter) Shutdown(context.Context) error {
	f.shutdown.Store(true)
	return nil
}

// fakeTarget is a target over fallback whose Set builds fake exporters, kept in made.
func fakeTarget(fallback *fakeExporter) (*Target, *[]*fakeExporter, *sync.Mutex) {
	var mu sync.Mutex
	made := []*fakeExporter{}
	t := NewTarget()
	t.newExporter = func(string, string) (sdktrace.SpanExporter, error) {
		mu.Lock()
		defer mu.Unlock()
		exp := &fakeExporter{}
		made = append(made, exp)
		return exp, nil
	}
	t.useFallback(fallback)
	return t, &made, &mu
}

// exportOne sends one span through t.
func exportOne(t *testing.T, target *Target) {
	t.Helper()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(target))
	_, span := tp.Tracer("test").Start(context.Background(), "request")
	span.End()
}

// Spans go where the config file says until a target is set, then to the target, nowhere
// when it says tracing off, and back where the config file says once cleared. Replaced
// exporters are shut down; the config file's only with the target.
func TestTargetSendsSpansWhereItIsTold(t *testing.T) {
	fallback := &fakeExporter{}
	target, made, mu := fakeTarget(fallback)

	exportOne(t, target)
	target.Set("http://collector-a:4319", "")
	exportOne(t, target)
	target.Set("http://collector-a:4319", "")
	target.Set("", "")
	exportOne(t, target)
	target.Clear()
	exportOne(t, target)

	mu.Lock()
	require.Len(t, *made, 1, "the same target twice builds one exporter")
	a := (*made)[0]
	mu.Unlock()
	assert.EqualValues(t, 2, fallback.spans.Load())
	assert.EqualValues(t, 1, a.spans.Load())
	assert.Eventually(t, a.shutdown.Load, time.Second, 5*time.Millisecond, "the replaced exporter is shut down")
	assert.False(t, fallback.shutdown.Load())

	require.NoError(t, target.Shutdown(context.Background()))
	assert.True(t, fallback.shutdown.Load())
	target.Set("http://collector-b:4319", "")
	mu.Lock()
	assert.Len(t, *made, 1, "a target set after shutdown")
	mu.Unlock()
}

// A change doesn't wait for an export that is running: that export finishes on its exporter,
// which is shut down only after it.
func TestTargetChangeDoesNotWaitForRunningExports(t *testing.T) {
	fallback := &fakeExporter{block: make(chan struct{}), started: make(chan struct{}, 1)}
	target, made, mu := fakeTarget(fallback)
	target.fallback = nil // the slow exporter is owned like a target's, to see when it is shut down
	target.current.Load().own = true

	done := make(chan error, 1)
	go func() { done <- target.ExportSpans(context.Background(), make([]sdktrace.ReadOnlySpan, 3)) }()
	<-fallback.started

	changed := make(chan struct{})
	go func() {
		target.Set("http://collector-a:4319", "")
		close(changed)
	}()
	select {
	case <-changed:
	case <-time.After(time.Second):
		t.Fatal("the change waited for a running export")
	}
	require.NoError(t, target.ExportSpans(context.Background(), make([]sdktrace.ReadOnlySpan, 2)))
	mu.Lock()
	assert.EqualValues(t, 2, (*made)[0].spans.Load(), "a new export goes to the new target")
	mu.Unlock()
	time.Sleep(50 * time.Millisecond)
	assert.False(t, fallback.shutdown.Load(), "shut down while its export ran")

	close(fallback.block)
	require.NoError(t, <-done)
	assert.EqualValues(t, 3, fallback.spans.Load())
	assert.Eventually(t, fallback.shutdown.Load, time.Second, 5*time.Millisecond)
}

// Spans made while the target keeps changing all reach an exporter: none is dropped.
func TestTargetChangesDropNoSpans(t *testing.T) {
	fallback := &fakeExporter{}
	target, made, mu := fakeTarget(fallback)
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(target, sdktrace.WithBatchTimeout(time.Millisecond),
		sdktrace.WithMaxQueueSize(100000)))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	const workers, perWorker = 8, 500
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				_, span := tp.Tracer("test").Start(context.Background(), "request")
				span.End()
			}
		}()
	}
	for i := range 50 {
		if i%5 == 4 {
			target.Clear()
		} else {
			target.Set("http://collector:4319", strconv.Itoa(i))
		}
		time.Sleep(time.Millisecond)
	}
	wg.Wait()
	require.NoError(t, tp.ForceFlush(context.Background()))

	total := fallback.spans.Load()
	mu.Lock()
	for _, exp := range *made {
		total += exp.spans.Load()
	}
	mu.Unlock()
	assert.EqualValues(t, workers*perWorker, total)
}

// An endpoint that is not http(s)://host:port keeps spans where they went; the key is never
// logged.
func TestTargetWithABadEndpointKeepsTheCurrentExporter(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	key := "test-" + rand.Text()
	fallback := &fakeExporter{}
	target := NewTarget()
	target.useFallback(fallback)

	for _, endpoint := range []string{"collector:4319", "ftp://collector:4319", "http://collector"} {
		target.Set(endpoint, key)
	}
	exportOne(t, target)
	assert.EqualValues(t, 1, fallback.spans.Load())
	assert.NotContains(t, logs.String(), key)

	target.Set("http://collector:4319", key)
	assert.NotContains(t, logs.String(), key)
	require.NoError(t, target.Shutdown(context.Background()))
}

// authCollector records each export's authorization header.
type authCollector struct {
	coltracepb.UnimplementedTraceServiceServer
	mu   sync.Mutex
	auth []string
}

func (c *authCollector) Export(ctx context.Context, _ *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	c.mu.Lock()
	c.auth = append(c.auth, strings.Join(md.Get("authorization"), ","))
	c.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func (c *authCollector) exports() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.auth...)
}

// serveCollector serves c on a local port and returns its address.
func serveCollector(t *testing.T, c *authCollector, opts ...grpc.ServerOption) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer(opts...)
	coltracepb.RegisterTraceServiceServer(srv, c)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// The target's exporter sends the target's key, never the config file's, and none when the
// target has none.
func TestTargetSendsItsKeyAndNotTheConfigFilesKey(t *testing.T) {
	configKey, key := "test-"+rand.Text(), "test-"+rand.Text()
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_HEADERS", "Authorization=Bearer "+configKey)
	coll := &authCollector{}
	addr := serveCollector(t, coll)

	target := NewTarget()
	target.useFallback(&fakeExporter{})
	t.Cleanup(func() { _ = target.Shutdown(context.Background()) })
	target.Set("http://"+addr, key)
	exportOne(t, target)
	target.Set("http://"+addr, "")
	exportOne(t, target)

	assert.Equal(t, []string{"Bearer " + key, ""}, coll.exports())
}

// selfSignedCert is a certificate for 127.0.0.1 made per run, and a file holding it as a CA.
func selfSignedCert(t *testing.T) (tls.Certificate, string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "collector"},
		NotBefore:             time.Now().Add(-time.Minute),
		NotAfter:              time.Now().Add(time.Hour),
		IPAddresses:           []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "ca.pem")
	require.NoError(t, os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600))
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}, file
}

// An https target trusts the CA the environment names, and an http target stays plaintext
// with that CA set.
func TestTargetUsesTheEnvironmentsCAForHTTPS(t *testing.T) {
	cert, caFile := selfSignedCert(t)
	t.Setenv("OTEL_EXPORTER_OTLP_TRACES_CERTIFICATE", caFile)
	overTLS, plain := &authCollector{}, &authCollector{}
	tlsAddr := serveCollector(t, overTLS, grpc.Creds(credentials.NewServerTLSFromCert(&cert)))
	plainAddr := serveCollector(t, plain)
	key := "test-" + rand.Text()

	target := NewTarget()
	target.useFallback(&fakeExporter{})
	t.Cleanup(func() { _ = target.Shutdown(context.Background()) })
	target.Set("https://"+tlsAddr, key)
	exportOne(t, target)
	target.Set("http://"+plainAddr, key)
	exportOne(t, target)

	assert.Equal(t, []string{"Bearer " + key}, overTLS.exports())
	assert.Equal(t, []string{"Bearer " + key}, plain.exports())
}
