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

package xdsclient

import (
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/tracing"
)

// recordingSink records what the client hands to the token sink.
type recordingSink struct {
	mu        sync.Mutex
	token     string
	expiresAt time.Time
	clears    int
}

func (s *recordingSink) Set(token string, expiresAt time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token, s.expiresAt = token, expiresAt
}

func (s *recordingSink) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.token, s.expiresAt = "", time.Time{}
	s.clears++
}

// tokenResource is the workload token as gateway-controller sends it on the wire.
func tokenResource(t *testing.T, token string, expiresAt time.Time) *anypb.Any {
	t.Helper()
	st, err := structpb.NewStruct(map[string]any{"token": token, "expiresAt": expiresAt.UTC().Format(time.RFC3339)})
	require.NoError(t, err)
	b, err := proto.Marshal(st)
	require.NoError(t, err)
	return &anypb.Any{TypeUrl: WorkloadTokenTypeURL, Value: b}
}

func newTokenClient(t *testing.T, sink WorkloadTokenSink) *Client {
	t.Helper()
	k, reg := createTestKernelAndRegistry(t)
	cfg := createValidTestConfig()
	cfg.WorkloadToken = sink
	client, err := NewClient(cfg, k, reg, resolver.DefaultRegistry())
	require.NoError(t, err)
	return client
}

func TestClient_HandleWorkloadToken(t *testing.T) {
	sink := &recordingSink{}
	client := newTokenClient(t, sink)
	expiresAt := time.Now().Add(15 * time.Minute).Truncate(time.Second)

	require.NoError(t, client.handleWorkloadToken([]*anypb.Any{tokenResource(t, "secret-token", expiresAt)}))
	assert.Equal(t, "secret-token", sink.token)
	assert.True(t, expiresAt.Equal(sink.expiresAt))

	require.NoError(t, client.handleWorkloadToken(nil))
	assert.Empty(t, sink.token)
	assert.Equal(t, 1, sink.clears)

	require.NoError(t, client.handleWorkloadToken([]*anypb.Any{tokenResource(t, "secret-token", expiresAt)}))
	empty, err := proto.Marshal(&structpb.Struct{})
	require.NoError(t, err)
	require.NoError(t, client.handleWorkloadToken([]*anypb.Any{{TypeUrl: WorkloadTokenTypeURL, Value: empty}}))
	assert.Empty(t, sink.token, "an empty token from the controller withdraws it")
	assert.Equal(t, 2, sink.clears)
}

func TestClient_HandleWorkloadToken_RejectsBadResourcesWithoutEchoingThem(t *testing.T) {
	sink := &recordingSink{}
	client := newTokenClient(t, sink)
	good := tokenResource(t, "secret-token", time.Now().Add(time.Minute))
	noExpiry, err := structpb.NewStruct(map[string]any{"token": "secret-token"})
	require.NoError(t, err)
	noExpiryBytes, err := proto.Marshal(noExpiry)
	require.NoError(t, err)

	for name, resources := range map[string][]*anypb.Any{
		"two tokens":   {good, good},
		"wrong type":   {{TypeUrl: APIKeyStateTypeURL, Value: good.GetValue()}},
		"no expiry":    {{TypeUrl: WorkloadTokenTypeURL, Value: noExpiryBytes}},
		"not a struct": {{TypeUrl: WorkloadTokenTypeURL, Value: []byte{0xff, 0xff}}},
	} {
		t.Run(name, func(t *testing.T) {
			err := client.handleWorkloadToken(resources)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), "secret-token")
		})
	}
	assert.Empty(t, sink.token)
}

func TestClient_HandleWorkloadToken_WithoutSinkIsUnexpected(t *testing.T) {
	client := newTokenClient(t, nil)
	err := client.handleDiscoveryResponse(&discoveryv3.DiscoveryResponse{
		TypeUrl:   WorkloadTokenTypeURL,
		Resources: []*anypb.Any{tokenResource(t, "secret-token", time.Now().Add(time.Minute))},
	})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "secret-token")
}

func TestClient_SendDiscoveryRequest_AsksForWorkloadTokenOnlyWithSink(t *testing.T) {
	for _, withSink := range []bool{false, true} {
		var sink WorkloadTokenSink
		if withSink {
			sink = &recordingSink{}
		}
		client := newTokenClient(t, sink)
		client.workloadTokenVersion = "7"
		stream := &mockADSStream{}
		client.stream = stream

		require.NoError(t, client.sendDiscoveryRequest("", ""))

		var tokenReqs []*discoveryv3.DiscoveryRequest
		for _, req := range stream.sentRequests {
			if req.GetTypeUrl() == WorkloadTokenTypeURL {
				tokenReqs = append(tokenReqs, req)
			}
		}
		if !withSink {
			assert.Empty(t, tokenReqs)
			continue
		}
		require.Len(t, tokenReqs, 1)
		assert.Empty(t, tokenReqs[0].GetVersionInfo(), "asks afresh on every connect")
	}
}

// tokenADSServer is a fake policy xDS server that sends each pushed token once the engine asks for it.
type tokenADSServer struct {
	discoveryv3.UnimplementedAggregatedDiscoveryServiceServer
	t    *testing.T
	push chan string
}

func (s *tokenADSServer) StreamAggregatedResources(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesServer) error {
	asked := make(chan struct{}, 1)
	go func() {
		for {
			req, err := stream.Recv()
			if err != nil {
				return
			}
			if req.GetTypeUrl() == WorkloadTokenTypeURL && req.GetResponseNonce() == "" {
				select {
				case asked <- struct{}{}:
				default:
				}
			}
		}
	}()
	select {
	case <-asked:
	case <-stream.Context().Done():
		return nil
	}
	for version := 1; ; version++ {
		select {
		case token := <-s.push:
			v := strconv.Itoa(version)
			if err := stream.Send(&discoveryv3.DiscoveryResponse{
				TypeUrl:     WorkloadTokenTypeURL,
				VersionInfo: v,
				Nonce:       v,
				Resources:   []*anypb.Any{tokenResource(s.t, token, time.Now().Add(15*time.Minute))},
			}); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

// otlpAuthRecorder is a fake OTLP collector that records each export's authorization header.
type otlpAuthRecorder struct {
	coltracepb.UnimplementedTraceServiceServer
	mu   sync.Mutex
	auth []string
}

func (r *otlpAuthRecorder) Export(ctx context.Context, _ *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	r.mu.Lock()
	r.auth = append(r.auth, strings.Join(md.Get("authorization"), ","))
	r.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func serveTest(t *testing.T, register func(*grpc.Server)) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	register(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// TestWorkloadToken_FromXDSToExportHeader runs the token from a fake controller through the xDS
// client into the span exporter, and has a fake collector record the header across a token change.
func TestWorkloadToken_FromXDSToExportHeader(t *testing.T) {
	ads := &tokenADSServer{t: t, push: make(chan string, 4)}
	adsAddr := serveTest(t, func(s *grpc.Server) { discoveryv3.RegisterAggregatedDiscoveryServiceServer(s, ads) })
	collector := &otlpAuthRecorder{}
	collectorAddr := serveTest(t, func(s *grpc.Server) { coltracepb.RegisterTraceServiceServer(s, collector) })

	token := tracing.NewWorkloadToken()
	shutdown, err := tracing.InitTracer(&config.Config{
		TracingConfig: config.TracingConfig{
			Enabled:            true,
			Endpoint:           collectorAddr,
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
	holds := func(want string) func() bool {
		return func() bool {
			md, err := token.GetRequestMetadata(context.Background())
			return err == nil && md["authorization"] == want
		}
	}

	k, reg := createTestKernelAndRegistry(t)
	cfg := createValidTestConfig()
	cfg.ServerAddress = adsAddr
	cfg.WorkloadToken = token
	client, err := NewClient(cfg, k, reg, resolver.DefaultRegistry())
	require.NoError(t, err)

	export()
	ads.push <- "token-1"
	require.NoError(t, client.Start())
	t.Cleanup(client.Stop)
	require.Eventually(t, holds("Bearer token-1"), 5*time.Second, 10*time.Millisecond)
	export()

	ads.push <- "token-2"
	require.Eventually(t, holds("Bearer token-2"), 5*time.Second, 10*time.Millisecond)
	export()

	collector.mu.Lock()
	defer collector.mu.Unlock()
	assert.Equal(t, []string{"", "Bearer token-1", "Bearer token-2"}, collector.auth)
}
