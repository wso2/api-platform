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

package policyxds

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discoverygrpc "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/apikeyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/subscriptionxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/workload"
)

// fakeClock is a settable clock for the publisher.
type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time { return c.t }

func newTestPublisher(logs *bytes.Buffer) (*WorkloadTokenPublisher, *fakeClock) {
	clock := &fakeClock{t: time.Now()}
	p := NewWorkloadTokenPublisher(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	p.now = clock.now
	return p, clock
}

// tokenOf reads the token from a cached Struct or from an Any sent on the wire.
func tokenOf(t *testing.T, res types.Resource) string {
	t.Helper()
	st, ok := res.(*structpb.Struct)
	if !ok {
		a, isAny := res.(*anypb.Any)
		require.True(t, isAny)
		require.Equal(t, WorkloadTokenTypeURL, a.GetTypeUrl())
		st = &structpb.Struct{}
		require.NoError(t, proto.Unmarshal(a.GetValue(), st))
	}
	return st.GetFields()["token"].GetStringValue()
}

func publishedToken(t *testing.T, p *WorkloadTokenPublisher) string {
	t.Helper()
	res, ok := p.cache.GetResources()[workloadTokenName]
	if !ok {
		return ""
	}
	return tokenOf(t, res)
}

func TestWorkloadTokenPublisher_SendsAgainOnlyPastHalfLife(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	start := clock.t
	src := workload.NewTokenProvider()

	// Sixteen minutes of 10-second heartbeats, each bringing a new 15-minute token.
	var sent []string
	for i := 0; i <= 96; i++ {
		clock.t = start.Add(time.Duration(i) * 10 * time.Second)
		src.Set(fmt.Sprintf("token-%d", i), clock.t.Add(15*time.Minute))
		p.refresh(src)
		if got := publishedToken(t, p); len(sent) == 0 || sent[len(sent)-1] != got {
			sent = append(sent, got)
		}
	}

	assert.Equal(t, []string{"token-0", "token-45", "token-90"}, sent)
	assert.NotContains(t, logs.String(), "token-")
}

func TestWorkloadTokenPublisher_WithdrawsWhenSourceHasNone(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	src := workload.NewTokenProvider()

	src.Set("secret-token", clock.t.Add(15*time.Minute))
	p.refresh(src)
	require.Equal(t, "secret-token", publishedToken(t, p))

	src.Clear()
	p.refresh(src)
	assert.Empty(t, publishedToken(t, p))
	assert.Len(t, p.cache.GetResources(), 1, "withdrawn as an empty token, which SotW can deliver")

	src.Set("next-token", clock.t.Add(15*time.Minute))
	p.refresh(src)
	assert.Equal(t, "next-token", publishedToken(t, p))
	assert.NotContains(t, logs.String(), "secret-token")
	assert.NotContains(t, logs.String(), "next-token")
}

func TestWorkloadTokenPublisher_RunFollowsSource(t *testing.T) {
	var logs bytes.Buffer
	p, _ := newTestPublisher(&logs)
	src := workload.NewTokenProvider()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		p.Run(ctx, src)
		close(done)
	}()

	src.Set("first-token", time.Now().Add(15*time.Minute))
	require.Eventually(t, func() bool { return publishedToken(t, p) == "first-token" }, 2*time.Second, 10*time.Millisecond)
	src.Clear()
	require.Eventually(t, func() bool { return publishedToken(t, p) == "" }, 2*time.Second, 10*time.Millisecond)

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after its context ended")
	}
}

func TestWorkloadTokenPublisher_StringRedactsToken(t *testing.T) {
	var logs bytes.Buffer
	p, clock := newTestPublisher(&logs)
	src := workload.NewTokenProvider()
	src.Set("secret-token", clock.t.Add(15*time.Minute))
	p.refresh(src)

	assert.NotContains(t, fmt.Sprint(p), "secret-token")
	assert.NotContains(t, fmt.Sprintf("%v %s", p, p), "secret-token")
}

func TestWorkloadTokenRouter_PicksCacheByType(t *testing.T) {
	rest := NewSnapshotManager(slog.Default()).GetPolicyCache()
	tokens := NewWorkloadTokenPublisher(nil).GetCache()
	r := workloadTokenRouter{rest: rest, tokens: tokens}

	assert.Equal(t, tokens, r.pick(WorkloadTokenTypeURL))
	assert.Equal(t, rest, r.pick(PolicyChainTypeURL))
	assert.Equal(t, rest, r.pick(RouteConfigTypeURL))
}

// TestServer_SendsWorkloadTokenOnConnectAndPastHalfLife drives the real policy xDS server over gRPC.
func TestServer_SendsWorkloadTokenOnConnectAndPastHalfLife(t *testing.T) {
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	s := NewServer(NewSnapshotManager(log), apikeyxds.NewAPIKeySnapshotManager(nil, log),
		lazyresourcexds.NewLazyResourceSnapshotManager(nil, log), subscriptionxds.NewSnapshotManager(nil, log), nil, 0, log)
	clock := &fakeClock{t: time.Now()}
	start := clock.t
	s.WorkloadTokens().now = clock.now

	src := workload.NewTokenProvider()
	src.Set("token-a", start.Add(15*time.Minute))
	s.WorkloadTokens().refresh(src)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = s.grpcServer.Serve(lis) }()
	t.Cleanup(s.grpcServer.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := discoverygrpc.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(ctx)
	require.NoError(t, err)

	responses := make(chan *discoverygrpc.DiscoveryResponse, 8)
	go func() {
		for {
			resp, err := stream.Recv()
			if err != nil {
				close(responses)
				return
			}
			responses <- resp
		}
	}()
	node := &core.Node{Id: "policy-engine"}
	next := func() *discoverygrpc.DiscoveryResponse {
		t.Helper()
		select {
		case resp, ok := <-responses:
			require.True(t, ok, "stream ended")
			return resp
		case <-time.After(5 * time.Second):
			t.Fatal("no response from the policy xDS server")
			return nil
		}
	}
	ack := func(resp *discoverygrpc.DiscoveryResponse) {
		require.NoError(t, stream.Send(&discoverygrpc.DiscoveryRequest{
			TypeUrl: WorkloadTokenTypeURL, VersionInfo: resp.GetVersionInfo(), ResponseNonce: resp.GetNonce(), Node: node,
		}))
	}

	// On connect the engine gets the token already held.
	require.NoError(t, stream.Send(&discoverygrpc.DiscoveryRequest{TypeUrl: WorkloadTokenTypeURL, Node: node}))
	resp := next()
	require.Len(t, resp.GetResources(), 1)
	assert.Equal(t, "token-a", tokenOf(t, resp.GetResources()[0]))
	ack(resp)

	// Heartbeats before half-life bring new tokens but send nothing.
	for i := 1; i <= 5; i++ {
		clock.t = start.Add(time.Duration(i) * 10 * time.Second)
		src.Set(fmt.Sprintf("token-hb-%d", i), clock.t.Add(15*time.Minute))
		s.WorkloadTokens().refresh(src)
	}
	select {
	case resp := <-responses:
		t.Fatalf("unexpected response before half-life: %d resources", len(resp.GetResources()))
	case <-time.After(300 * time.Millisecond):
	}

	// Past half-life the newest token is sent.
	clock.t = start.Add(8 * time.Minute)
	src.Set("token-b", clock.t.Add(15*time.Minute))
	s.WorkloadTokens().refresh(src)
	resp = next()
	require.Len(t, resp.GetResources(), 1)
	assert.Equal(t, "token-b", tokenOf(t, resp.GetResources()[0]))
	ack(resp)

	// A cleared token reaches the engine as an empty one.
	src.Clear()
	s.WorkloadTokens().refresh(src)
	resp = next()
	require.Len(t, resp.GetResources(), 1)
	assert.Empty(t, tokenOf(t, resp.GetResources()[0]))
}

// TestServer_ServesEmptyWorkloadTokenWhenOff keeps the stream open for an engine that asks while sharing is off.
func TestServer_ServesEmptyWorkloadTokenWhenOff(t *testing.T) {
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	s := NewServer(NewSnapshotManager(log), apikeyxds.NewAPIKeySnapshotManager(nil, log),
		lazyresourcexds.NewLazyResourceSnapshotManager(nil, log), subscriptionxds.NewSnapshotManager(nil, log), nil, 0, log)

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = s.grpcServer.Serve(lis) }()
	t.Cleanup(s.grpcServer.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	stream, err := discoverygrpc.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(ctx)
	require.NoError(t, err)

	require.NoError(t, stream.Send(&discoverygrpc.DiscoveryRequest{TypeUrl: WorkloadTokenTypeURL, Node: &core.Node{Id: "policy-engine"}}))
	resp, err := stream.Recv()
	require.NoError(t, err)
	assert.Equal(t, WorkloadTokenTypeURL, resp.GetTypeUrl())
	assert.Empty(t, resp.GetResources())
}
