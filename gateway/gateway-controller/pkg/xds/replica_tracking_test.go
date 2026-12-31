/*
 * Copyright (c) 2026, Choreo Labs LLC. (https://choreolabs.com).
 *
 * Choreo Labs licenses this file to you under the Apache License,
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

package xds

import (
	"context"
	"net"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/resource/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xdsstatus"
)

// testRouter is an Envoy as the controller sees it: one ADS stream.
type testRouter struct {
	t      *testing.T
	stream discovery.AggregatedDiscoveryService_StreamAggregatedResourcesClient
	close  func()
}

func connectRouter(t *testing.T, addr, replicaName string) *testRouter {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	stream, err := discovery.NewAggregatedDiscoveryServiceClient(conn).StreamAggregatedResources(ctx)
	require.NoError(t, err)
	r := &testRouter{t: t, stream: stream, close: func() { cancel(); _ = conn.Close() }}
	t.Cleanup(r.close)

	node := &core.Node{Id: "router-node", Cluster: "gateway-cluster"}
	if replicaName != "" {
		node.Metadata = &structpb.Struct{Fields: map[string]*structpb.Value{
			xdsstatus.ReplicaNameMetadataKey: structpb.NewStringValue(replicaName),
		}}
	}
	r.send(&discovery.DiscoveryRequest{Node: node, TypeUrl: resource.ClusterType})
	return r
}

func (r *testRouter) send(req *discovery.DiscoveryRequest) {
	r.t.Helper()
	require.NoError(r.t, r.stream.Send(req))
}

func (r *testRouter) receive() *discovery.DiscoveryResponse {
	r.t.Helper()
	resp, err := r.stream.Recv()
	require.NoError(r.t, err)
	return resp
}

func (r *testRouter) accept(resp *discovery.DiscoveryResponse) {
	r.t.Helper()
	r.send(&discovery.DiscoveryRequest{TypeUrl: resp.TypeUrl, VersionInfo: resp.VersionInfo, ResponseNonce: resp.Nonce})
}

func (r *testRouter) reject(resp *discovery.DiscoveryResponse, accepted string) {
	r.t.Helper()
	r.send(&discovery.DiscoveryRequest{TypeUrl: resp.TypeUrl, VersionInfo: accepted, ResponseNonce: resp.Nonce,
		ErrorDetail: status.New(codes.Internal, "regex program size too large").Proto()})
}

func eventuallyState(t *testing.T, tracker *xdsstatus.Tracker, replica string, want xdsstatus.State) {
	t.Helper()
	require.Eventually(t, func() bool {
		for _, r := range tracker.Replicas() {
			if r.Name == replica && r.State == want {
				return true
			}
		}
		return false
	}, 5*time.Second, 5*time.Millisecond, "replica %s should become %s; have %+v", replica, want, tracker.Replicas())
}

// Every Router shares one node ID, which is the key its snapshot is stored under. Naming the
// replicas must leave that so: a Router that gets no snapshot serves nothing.
func TestReplicasShareTheSnapshotAndAreTrackedApart(t *testing.T) {
	metrics.Init()
	store := storage.NewConfigStore()
	require.NoError(t, store.Add(makeRestAPI("uuid-1", "api-one", "/one")))
	sm, err := NewSnapshotManager(store, createTestLogger(), testRouterConfig(), nil, testConfig())
	require.NoError(t, err)
	require.NoError(t, sm.UpdateSnapshot(context.Background(), ""))

	tracker := xdsstatus.NewTracker(createTestLogger())
	srv := NewServer(sm, nil, 0, createTestLogger(), nil, WithReplicaTracker(tracker))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.grpcServer.Serve(ln) }()
	t.Cleanup(srv.grpcServer.Stop)

	const oldRuntime = "127.0.0.1" // sends no name, so it goes by its address
	healthy := connectRouter(t, ln.Addr().String(), "pod-healthy")
	slow := connectRouter(t, ln.Addr().String(), "pod-slow")
	rejecting := connectRouter(t, ln.Addr().String(), "pod-rejecting")
	old := connectRouter(t, ln.Addr().String(), "")

	var first string
	for _, r := range []*testRouter{healthy, slow, rejecting, old} {
		resp := r.receive()
		assert.NotEmpty(t, resp.Resources, "every Router gets the clusters")
		if first == "" {
			first = resp.VersionInfo
		}
		assert.Equal(t, first, resp.VersionInfo, "from the one shared snapshot")
		r.accept(resp)
	}
	for _, name := range []string{"pod-healthy", "pod-slow", "pod-rejecting", oldRuntime} {
		eventuallyState(t, tracker, name, xdsstatus.StateInSync)
	}

	require.NoError(t, store.Add(makeRestAPI("uuid-2", "api-two", "/two")))
	require.NoError(t, sm.UpdateSnapshot(context.Background(), ""))
	healthy.accept(healthy.receive())
	old.accept(old.receive())
	unanswered := slow.receive()
	rejecting.reject(rejecting.receive(), first)

	eventuallyState(t, tracker, "pod-healthy", xdsstatus.StateInSync)
	eventuallyState(t, tracker, oldRuntime, xdsstatus.StateInSync)
	eventuallyState(t, tracker, "pod-slow", xdsstatus.StateUpdating)
	eventuallyState(t, tracker, "pod-rejecting", xdsstatus.StateRejected)

	slow.accept(unanswered)
	eventuallyState(t, tracker, "pod-slow", xdsstatus.StateInSync)

	slow.close()
	eventuallyState(t, tracker, "pod-slow", xdsstatus.StateDisconnected)
	back := connectRouter(t, ln.Addr().String(), "pod-slow")
	back.accept(back.receive())
	eventuallyState(t, tracker, "pod-slow", xdsstatus.StateInSync)
}

func TestClosedStreamLeavesNoNonceBehind(t *testing.T) {
	metrics.Init()
	cb := NewServerCallbacks(createTestLogger(), nil, nil)
	cb.OnStreamResponse(context.Background(), 1, nil, &discovery.DiscoveryResponse{Nonce: "1"})
	cb.OnStreamClosed(1, nil)
	assert.Empty(t, cb.pendingNonces)
}
