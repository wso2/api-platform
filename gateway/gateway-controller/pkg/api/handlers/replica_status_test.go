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

package handlers

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"testing"

	core "github.com/envoyproxy/go-control-plane/envoy/config/core/v3"
	discovery "github.com/envoyproxy/go-control-plane/envoy/service/discovery/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	adminapi "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/admin"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/xdsstatus"
)

func TestGetXDSSyncStatusNamesTheReplicaThatIsNotUpToDate(t *testing.T) {
	metrics.Init()
	server := createTestAPIServer()
	tracker := xdsstatus.NewTracker(slog.New(slog.DiscardHandler))
	server.SetReplicaTracker(tracker)

	const typeURL = "type.googleapis.com/envoy.config.route.v3.RouteConfiguration"
	for id, name := range []string{"pod-a", "pod-b"} {
		tracker.StreamOpened(context.Background(), xdsstatus.ServerMain, int64(id))
		tracker.Request(xdsstatus.ServerMain, int64(id), &discovery.DiscoveryRequest{TypeUrl: typeURL, Node: &core.Node{
			Metadata: &structpb.Struct{Fields: map[string]*structpb.Value{"replica_name": structpb.NewStringValue(name)}}}})
		tracker.Response(xdsstatus.ServerMain, int64(id), &discovery.DiscoveryResponse{TypeUrl: typeURL, VersionInfo: "4", Nonce: "1"})
	}
	tracker.Request(xdsstatus.ServerMain, 0, &discovery.DiscoveryRequest{TypeUrl: typeURL, VersionInfo: "4", ResponseNonce: "1"})

	w, r := createTestContext("GET", "/xds_sync_status", nil)
	server.GetXDSSyncStatus(w, r)
	require.Equal(t, http.StatusOK, w.Code)

	var body adminapi.XDSSyncStatusResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	assert.NotEmpty(t, *body.Controller)
	replicas := *body.Replicas
	require.Len(t, replicas, 2)
	assert.Equal(t, "pod-a", replicas[0].Name)
	assert.Equal(t, adminapi.InSync, replicas[0].State)
	assert.Nil(t, replicas[0].BehindSince)
	assert.Equal(t, "4", *replicas[0].Resources[0].AcceptedVersion)
	assert.Equal(t, "pod-b", replicas[1].Name)
	assert.Equal(t, adminapi.Updating, replicas[1].State)
	assert.NotNil(t, replicas[1].BehindSince)
	assert.Nil(t, replicas[1].Resources[0].AcceptedVersion)
	assert.Nil(t, replicas[1].DisconnectedAt)
}

func TestGetXDSSyncStatusWithoutReplicasListsNone(t *testing.T) {
	w, r := createTestContext("GET", "/xds_sync_status", nil)
	createTestAPIServer().GetXDSSyncStatus(w, r)
	assert.Contains(t, w.Body.String(), `"replicas":[]`)
}
