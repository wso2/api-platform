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
	"crypto/rand"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/config"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/resolver"
	"github.com/wso2/api-platform/gateway/gateway-runtime/policy-engine/internal/tracing"
)

// targetSink records what the client hands it, and passes it on to next when set.
type targetSink struct {
	mu     sync.Mutex
	got    [][2]string
	clears int
	calls  atomic.Int32
	next   TracingTargetSink
}

func (s *targetSink) Set(endpoint, token string) {
	s.mu.Lock()
	s.got = append(s.got, [2]string{endpoint, token})
	s.mu.Unlock()
	if s.next != nil {
		s.next.Set(endpoint, token)
	}
	s.calls.Add(1)
}

func (s *targetSink) Clear() {
	s.mu.Lock()
	s.clears++
	s.mu.Unlock()
	if s.next != nil {
		s.next.Clear()
	}
	s.calls.Add(1)
}

// targetResource is a tracing target as gateway-controller sends it on the wire.
func targetResource(t *testing.T, endpoint, token string) *anypb.Any {
	t.Helper()
	st, err := structpb.NewStruct(map[string]any{"endpoint": endpoint, "token": token})
	require.NoError(t, err)
	b, err := proto.Marshal(st)
	require.NoError(t, err)
	return &anypb.Any{TypeUrl: TracingTargetTypeURL, Value: b}
}

func newTargetClient(t *testing.T, sink TracingTargetSink) *Client {
	t.Helper()
	k, reg := createTestKernelAndRegistry(t)
	cfg := createValidTestConfig()
	cfg.TracingTarget = sink
	client, err := NewClient(cfg, k, reg, resolver.DefaultRegistry())
	require.NoError(t, err)
	return client
}

// testKey is a stand-in gateway key, made per run.
func testKey() string { return "test-" + rand.Text() }

func TestClient_HandleTracingTarget(t *testing.T) {
	key := testKey()
	sink := &targetSink{}
	client := newTargetClient(t, sink)

	require.NoError(t, client.handleTracingTarget([]*anypb.Any{targetResource(t, "http://otel-collector:4319", key)}))
	require.NoError(t, client.handleTracingTarget([]*anypb.Any{targetResource(t, "", "")}))
	require.NoError(t, client.handleTracingTarget(nil))

	assert.Equal(t, [][2]string{{"http://otel-collector:4319", key}}, sink.got)
	assert.Equal(t, 2, sink.clears, "no endpoint and no resource go back to the config file")
}

func TestClient_HandleTracingTarget_RejectsBadResourcesWithoutEchoingThem(t *testing.T) {
	key := testKey()
	sink := &targetSink{}
	client := newTargetClient(t, sink)
	good := targetResource(t, "http://otel-collector:4319", key)

	for name, resources := range map[string][]*anypb.Any{
		"two targets":  {good, good},
		"wrong type":   {{TypeUrl: APIKeyStateTypeURL, Value: good.GetValue()}},
		"not a struct": {{TypeUrl: TracingTargetTypeURL, Value: append([]byte{0xff}, good.GetValue()...)}},
	} {
		err := client.handleTracingTarget(resources)
		require.Error(t, err, name)
		assert.NotContains(t, err.Error(), key, name)
	}
	assert.Empty(t, sink.got)
}

// The tracing target stream asks with no version, ACKs a target with its version and NACKs a
// bad one with the last good version; the policy stream never asks for it.
func TestClient_TracingTargetStream_AsksAfreshAndAcks(t *testing.T) {
	key := testKey()
	sink := &targetSink{}
	client := newTargetClient(t, sink)
	good := targetResource(t, "http://otel-collector:4319", key)
	stream := &mockADSStream{recvResponses: []*discoveryv3.DiscoveryResponse{
		{TypeUrl: TracingTargetTypeURL, VersionInfo: "1", Nonce: "a", Resources: []*anypb.Any{good}},
		{TypeUrl: TracingTargetTypeURL, VersionInfo: "2", Nonce: "b", Resources: []*anypb.Any{good, good}},
	}}

	require.ErrorIs(t, client.processTracingTargetStream(stream), io.EOF)

	var sent [][3]string
	for _, req := range stream.sentRequests {
		sent = append(sent, [3]string{req.GetTypeUrl(), req.GetVersionInfo(), req.GetResponseNonce()})
	}
	assert.Equal(t, [][3]string{
		{TracingTargetTypeURL, "", ""}, {TracingTargetTypeURL, "1", "a"}, {TracingTargetTypeURL, "1", "b"},
	}, sent)
	assert.Equal(t, [][2]string{{"http://otel-collector:4319", key}}, sink.got)

	policy := &mockADSStream{}
	client.stream = policy
	require.NoError(t, client.sendDiscoveryRequest("", ""))
	for _, req := range policy.sentRequests {
		assert.NotEqual(t, TracingTargetTypeURL, req.GetTypeUrl())
	}
}

// refusingADSServer serves policy chains, and ends any stream that asks for the tracing target
// as a controller that doesn't serve it does. Each send on again pushes a new policy chain
// version on the policy stream.
type refusingADSServer struct {
	discoveryv3.UnimplementedAggregatedDiscoveryServiceServer
	again         chan struct{}
	policyStreams atomic.Int32
	refused       atomic.Int32
}

func (s *refusingADSServer) StreamAggregatedResources(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesServer) error {
	reqs := make(chan *discoveryv3.DiscoveryRequest)
	go func() {
		for {
			req, err := stream.Recv()
			if err != nil {
				return
			}
			select {
			case reqs <- req:
			case <-stream.Context().Done():
				return
			}
		}
	}()
	var again chan struct{}
	version := 0
	push := func() error {
		version++
		v := strconv.Itoa(version)
		return stream.Send(&discoveryv3.DiscoveryResponse{TypeUrl: PolicyChainTypeURL, VersionInfo: v, Nonce: v})
	}
	for {
		select {
		case req := <-reqs:
			switch {
			case req.GetTypeUrl() == TracingTargetTypeURL:
				s.refused.Add(1)
				return status.Error(codes.Unknown, "unsupported combined cache type")
			case req.GetTypeUrl() == PolicyChainTypeURL && req.GetResponseNonce() == "":
				s.policyStreams.Add(1)
				again = s.again
				if err := push(); err != nil {
					return err
				}
			}
		case <-again:
			if err := push(); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

// A controller that doesn't serve the tracing target ends only the stream that asks for it:
// the policy stream stays open and keeps taking updates, and the target isn't asked for
// again on that connection.
func TestTracingTarget_ARefusingControllerLeavesTheOtherTypesWorking(t *testing.T) {
	for _, withSink := range []bool{false, true} {
		ads := &refusingADSServer{again: make(chan struct{})}
		addr := serveGRPC(t, func(s *grpc.Server) { discoveryv3.RegisterAggregatedDiscoveryServiceServer(s, ads) })
		sink := &targetSink{}
		k, reg := createTestKernelAndRegistry(t)
		cfg := createValidTestConfig()
		cfg.ServerAddress = addr
		if withSink {
			cfg.TracingTarget = sink
		}
		client, err := NewClient(cfg, k, reg, resolver.DefaultRegistry())
		require.NoError(t, err)
		require.NoError(t, client.Start())
		atVersion := func(v string) func() bool { return func() bool { return client.GetPolicyChainVersion() == v } }

		require.Eventually(t, atVersion("1"), 5*time.Second, 10*time.Millisecond)
		if withSink {
			require.Eventually(t, func() bool { return ads.refused.Load() == 1 }, 5*time.Second, 10*time.Millisecond)
		}
		select {
		case ads.again <- struct{}{}:
		case <-time.After(5 * time.Second):
			t.Fatal("the policy stream is gone")
		}
		require.Eventually(t, atVersion("2"), 5*time.Second, 10*time.Millisecond)
		assert.True(t, client.ConnectionStatus().Connected)
		assert.Equal(t, int32(1), ads.policyStreams.Load(), "the policy stream was never ended")
		wantRefused := int32(0)
		if withSink {
			wantRefused = 1
		}
		assert.Equal(t, wantRefused, ads.refused.Load())
		assert.Zero(t, sink.calls.Load())
		client.Stop()
	}
}

// targetADSServer is a fake policy xDS server that sends each pushed list of targets once the
// engine asks for them.
type targetADSServer struct {
	discoveryv3.UnimplementedAggregatedDiscoveryServiceServer
	push chan []*anypb.Any
}

func (s *targetADSServer) StreamAggregatedResources(stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesServer) error {
	asked := make(chan struct{}, 1)
	go func() {
		for {
			req, err := stream.Recv()
			if err != nil {
				return
			}
			if req.GetTypeUrl() == TracingTargetTypeURL && req.GetResponseNonce() == "" {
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
		case resources := <-s.push:
			v := strconv.Itoa(version)
			if err := stream.Send(&discoveryv3.DiscoveryResponse{
				TypeUrl: TracingTargetTypeURL, VersionInfo: v, Nonce: v, Resources: resources,
			}); err != nil {
				return err
			}
		case <-stream.Context().Done():
			return nil
		}
	}
}

// collector is a fake OTLP collector that records each export's authorization header.
type collector struct {
	coltracepb.UnimplementedTraceServiceServer
	mu   sync.Mutex
	auth []string
}

func (c *collector) Export(ctx context.Context, _ *coltracepb.ExportTraceServiceRequest) (*coltracepb.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	c.mu.Lock()
	c.auth = append(c.auth, strings.Join(md.Get("authorization"), ","))
	c.mu.Unlock()
	return &coltracepb.ExportTraceServiceResponse{}, nil
}

func (c *collector) exports() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.auth...)
}

func serveGRPC(t *testing.T, register func(*grpc.Server)) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := grpc.NewServer()
	register(srv)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// TestTracingTarget_FromXDSToExporter runs tracing targets from a fake controller through the
// xDS client into the span exporter: spans go where the config file says until a target
// comes, then to the target with its key, and back where the config file says, dropping
// none, once a target names no endpoint or there is no target.
func TestTracingTarget_FromXDSToExporter(t *testing.T) {
	ads := &targetADSServer{push: make(chan []*anypb.Any, 4)}
	adsAddr := serveGRPC(t, func(s *grpc.Server) { discoveryv3.RegisterAggregatedDiscoveryServiceServer(s, ads) })
	fromConfig, fromTarget := &collector{}, &collector{}
	configAddr := serveGRPC(t, func(s *grpc.Server) { coltracepb.RegisterTraceServiceServer(s, fromConfig) })
	targetAddr := serveGRPC(t, func(s *grpc.Server) { coltracepb.RegisterTraceServiceServer(s, fromTarget) })

	target := tracing.NewTarget()
	shutdown, err := tracing.InitTracerWithTarget(&config.Config{
		TracingConfig: config.TracingConfig{
			Enabled: true, Endpoint: configAddr, Insecure: true,
			BatchTimeout: time.Hour, MaxExportBatchSize: 512, SamplingRate: 1.0,
		},
	}, target)
	require.NoError(t, err)
	t.Cleanup(shutdown)
	tp, ok := otel.GetTracerProvider().(*sdktrace.TracerProvider)
	require.True(t, ok)
	export := func() {
		_, span := tp.Tracer("test").Start(context.Background(), "request")
		span.End()
		require.NoError(t, tp.ForceFlush(context.Background()))
	}

	sink := &targetSink{next: target}
	k, reg := createTestKernelAndRegistry(t)
	cfg := createValidTestConfig()
	cfg.ServerAddress = adsAddr
	cfg.TracingTarget = sink
	client, err := NewClient(cfg, k, reg, resolver.DefaultRegistry())
	require.NoError(t, err)

	export()
	key := testKey()
	ads.push <- []*anypb.Any{targetResource(t, "http://"+targetAddr, key)}
	require.NoError(t, client.Start())
	t.Cleanup(client.Stop)
	handed := func(n int32) func() bool { return func() bool { return sink.calls.Load() >= n } }
	require.Eventually(t, handed(1), 5*time.Second, 10*time.Millisecond)
	export()

	ads.push <- []*anypb.Any{targetResource(t, "", "")}
	require.Eventually(t, handed(2), 5*time.Second, 10*time.Millisecond)
	export()

	ads.push <- nil
	require.Eventually(t, handed(3), 5*time.Second, 10*time.Millisecond)
	export()

	assert.Equal(t, []string{"", "", ""}, fromConfig.exports(), "before the target, with no endpoint and with none")
	assert.Equal(t, []string{"Bearer " + key}, fromTarget.exports(), "with the target")
}
