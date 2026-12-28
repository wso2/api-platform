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

package policyxds

import (
	"context"
	"log/slog"
	"net"
	"testing"
	"time"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/envoyproxy/go-control-plane/pkg/cache/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/apikeyxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/lazyresourcexds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/subscriptionxds"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xdsstatus"
)

func startTrackedServer(t *testing.T) (*SnapshotManager, *xdsstatus.Tracker, discovery.AggregatedDiscoveryServiceClient) {
	t.Helper()
	metrics.Init()
	log := slog.New(slog.DiscardHandler)
	sm := NewSnapshotManager(log)
	tracker := xdsstatus.NewTracker(log)
	srv := NewServer(sm,
		apikeyxds.NewAPIKeySnapshotManager(storage.NewAPIKeyStore(log), log),
		lazyresourcexds.NewLazyResourceSnapshotManager(storage.NewLazyResourceStore(log), log),
		subscriptionxds.NewSnapshotManager(nil, log), nil, 0, log, WithReplicaTracker(tracker))
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.grpcServer.Serve(ln) }()
	t.Cleanup(srv.grpcServer.Stop)
	conn, err := grpc.NewClient(ln.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return sm, tracker, discovery.NewAggregatedDiscoveryServiceClient(conn)
}

func onlyReplica(t *testing.T, tracker *xdsstatus.Tracker, want xdsstatus.State) xdsstatus.ReplicaStatus {
	t.Helper()
	require.Eventually(t, func() bool {
		r := tracker.Replicas()
		return len(r) == 1 && r[0].State == want
	}, 5*time.Second, 5*time.Millisecond, "want %s, have %+v", want, tracker.Replicas())
	return tracker.Replicas()[0]
}

// A policy engine that predates error details rejects an update by answering with the
// version it kept. The linear cache takes that as an answer and sends nothing more, so the
// engine stays on its old policies until something else changes.
func TestOldPolicyEngineRejectionIsNotTakenAsAccepted(t *testing.T) {
	sm, tracker, client := startTrackedServer(t)
	marker, err := buildDeletionMarkerResource("route")
	require.NoError(t, err)
	sm.policyCache.SetResources(map[string]types.Resource{"route": marker})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream, err := client.StreamAggregatedResources(ctx)
	require.NoError(t, err)
	node := &core.Node{Id: "policy-engine", Cluster: "policy-engine-cluster"}
	send := func(version, nonce string) {
		require.NoError(t, stream.Send(&discovery.DiscoveryRequest{Node: node, TypeUrl: PolicyChainTypeURL, VersionInfo: version, ResponseNonce: nonce}))
	}
	send("", "")
	resp, err := stream.Recv()
	require.NoError(t, err)
	accepted := resp.VersionInfo
	send(accepted, resp.Nonce)
	onlyReplica(t, tracker, xdsstatus.StateInSync)

	sm.policyCache.SetResources(map[string]types.Resource{"route": marker})
	resp, err = stream.Recv()
	require.NoError(t, err)
	send(accepted, resp.Nonce)
	r := onlyReplica(t, tracker, xdsstatus.StateRejected)
	assert.Equal(t, xdsstatus.ComponentPolicyEngine, r.Component)
	assert.Equal(t, accepted, r.Resources[0].AcceptedVersion)
	assert.Equal(t, resp.VersionInfo, r.Resources[0].RejectedVersion)
}

// Removing the last event channel raises the cache version without sending a response.
// Comparing versions would then show a healthy event gateway as behind for good.
func TestCacheVersionWithoutAResponseIsNotBehind(t *testing.T) {
	sm, tracker, client := startTrackedServer(t)
	marker, err := buildDeletionMarkerResource("channel")
	require.NoError(t, err)
	sm.eventChannelCache.SetResources(map[string]types.Resource{"channel": marker})

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	stream, err := client.StreamAggregatedResources(ctx)
	require.NoError(t, err)
	node := &core.Node{Id: "event-gateway-node", Cluster: "event-gateway"}
	require.NoError(t, stream.Send(&discovery.DiscoveryRequest{Node: node, TypeUrl: EventChannelConfigTypeURL}))
	resp, err := stream.Recv()
	require.NoError(t, err)
	require.NoError(t, stream.Send(&discovery.DiscoveryRequest{Node: node, TypeUrl: EventChannelConfigTypeURL, VersionInfo: resp.VersionInfo, ResponseNonce: resp.Nonce}))
	onlyReplica(t, tracker, xdsstatus.StateInSync)

	sm.eventChannelCache.SetResources(nil)
	time.Sleep(200 * time.Millisecond)
	r := onlyReplica(t, tracker, xdsstatus.StateInSync)
	assert.Equal(t, xdsstatus.ComponentEventGateway, r.Component)
	assert.Equal(t, resp.VersionInfo, r.Resources[0].SentVersion, "nothing more was sent")
}
