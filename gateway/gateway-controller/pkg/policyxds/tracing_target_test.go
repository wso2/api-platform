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
	"crypto/rand"
	"errors"
	"log/slog"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	discoveryv3 "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/v3"
	"github.com/envoyproxy/go-control-plane/pkg/server/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
)

// testTracingToken is a stand-in key, made per run.
var testTracingToken = "test-" + rand.Text()

// watchedCache records the type of the last watch it was asked for.
type watchedCache struct {
	watched atomic.Value
}

func (c *watchedCache) CreateWatch(req *cache.Request, _ cache.Subscription, _ chan cache.Response) (func(), error) {
	c.watched.Store(req.GetTypeUrl())
	return func() {}, nil
}

func (c *watchedCache) CreateDeltaWatch(req *cache.DeltaRequest, _ cache.Subscription, _ chan cache.DeltaResponse) (func(), error) {
	c.watched.Store(req.GetTypeUrl())
	return func() {}, nil
}

func (c *watchedCache) Fetch(context.Context, *cache.Request) (cache.Response, error) {
	return nil, errors.New("not served")
}

// tracingTargetStream serves router over a real ADS stream and returns a client stream to it.
func tracingTargetStream(t *testing.T, router tracingTargetRouter) discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	grpcServer := grpc.NewServer()
	discoveryv3.RegisterAggregatedDiscoveryServiceServer(grpcServer, server.NewServer(ctx, router, server.CallbackFuncs{}))
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)

	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	stream, err := discoveryv3.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(ctx)
	require.NoError(t, err)
	return stream
}

// recvTarget reads the next response and returns its targets as endpoint/token pairs.
func recvTarget(t *testing.T, stream discoveryv3.AggregatedDiscoveryService_StreamAggregatedResourcesClient) (*discoveryv3.DiscoveryResponse, [][2]string) {
	t.Helper()
	got := make(chan *discoveryv3.DiscoveryResponse, 1)
	errs := make(chan error, 1)
	go func() {
		resp, err := stream.Recv()
		if err != nil {
			errs <- err
			return
		}
		got <- resp
	}()
	select {
	case err := <-errs:
		require.NoError(t, err)
	case resp := <-got:
		require.Equal(t, TracingTargetTypeURL, resp.GetTypeUrl())
		var targets [][2]string
		for _, res := range resp.GetResources() {
			require.Equal(t, TracingTargetTypeURL, res.GetTypeUrl())
			st := &structpb.Struct{}
			require.NoError(t, proto.Unmarshal(res.GetValue(), st))
			targets = append(targets, [2]string{st.GetFields()["endpoint"].GetStringValue(), st.GetFields()["token"].GetStringValue()})
		}
		return resp, targets
	case <-time.After(5 * time.Second):
		t.Fatal("no tracing target response")
	}
	return nil, nil
}

// The policy engine gets nothing until the control plane says where spans go, then each
// change, over its stream; other types still come from the rest of the caches.
func TestTracingTargetIsServedOverThePolicyStream(t *testing.T) {
	var logs bytes.Buffer
	publisher := NewTracingTargetPublisher(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	rest := &watchedCache{}
	stream := tracingTargetStream(t, tracingTargetRouter{rest: rest, targets: publisher.GetCache()})

	require.NoError(t, stream.Send(&discoveryv3.DiscoveryRequest{TypeUrl: TracingTargetTypeURL}))
	resp, targets := recvTarget(t, stream)
	assert.Empty(t, targets, "a target before the control plane sent one")

	ack := func(resp *discoveryv3.DiscoveryResponse) {
		require.NoError(t, stream.Send(&discoveryv3.DiscoveryRequest{
			TypeUrl: TracingTargetTypeURL, VersionInfo: resp.GetVersionInfo(), ResponseNonce: resp.GetNonce(),
		}))
	}
	ack(resp)
	require.NoError(t, publisher.Set("http://otel-collector:4319", testTracingToken))
	resp, targets = recvTarget(t, stream)
	assert.Equal(t, [][2]string{{"http://otel-collector:4319", testTracingToken}}, targets)

	ack(resp)
	require.NoError(t, publisher.Set("", ""))
	_, targets = recvTarget(t, stream)
	assert.Equal(t, [][2]string{{"", ""}}, targets, "tracing off")

	require.NoError(t, stream.Send(&discoveryv3.DiscoveryRequest{TypeUrl: PolicyChainTypeURL}))
	assert.Eventually(t, func() bool { return rest.watched.Load() == PolicyChainTypeURL }, 5*time.Second, 10*time.Millisecond)
	assert.NotContains(t, logs.String(), testTracingToken)
	assert.NotContains(t, publisher.String(), testTracingToken)
}

// Setting the same target again sends nothing new.
func TestTracingTargetUnchangedIsNotSentAgain(t *testing.T) {
	var logs bytes.Buffer
	publisher := NewTracingTargetPublisher(slog.New(slog.NewTextHandler(&logs, nil)))
	require.NoError(t, publisher.Set("https://collector.example.com:4319", testTracingToken))
	require.NoError(t, publisher.Set("https://collector.example.com:4319", testTracingToken))
	assert.Equal(t, 1, strings.Count(logs.String(), "Sent the policy engine where to send its spans"))
	require.NoError(t, publisher.Set("https://collector.example.com:4319", testTracingToken+"-2"))
	assert.Equal(t, 2, strings.Count(logs.String(), "Sent the policy engine where to send its spans"))
	assert.NotContains(t, logs.String(), testTracingToken)
}
