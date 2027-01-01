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

package controlplane

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

func saveTestAgent(t *testing.T, db storage.Storage, uuid, cpArtifactID, handle string) {
	t.Helper()
	upstream := "https://weather.internal/a2a"
	agent := api.AgentConfiguration{
		ApiVersion: api.AgentConfigurationApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.AgentConfigurationKindAgent,
		Metadata:   api.Metadata{Name: handle},
		Spec: api.AgentConfigData{
			DisplayName: handle, Version: "v1.0",
			Upstream: api.AgentConfigData_Upstream{Url: &upstream},
			A2a:      api.A2AConfig{ProtocolVersion: "1.0"},
		},
	}
	require.NoError(t, db.SaveConfig(&models.StoredConfig{
		UUID: uuid, CPArtifactID: cpArtifactID, Kind: models.KindAgent, Handle: handle, DisplayName: handle,
		Version: "v1.0", SourceConfiguration: agent, Configuration: agent, DesiredState: models.StateDeployed,
	}))
}

// The bulk sync covers Agents: the control plane's list replaces the local one, and an Agent the
// control plane can't answer for keeps its subscriptions.
func TestClient_syncSubscriptionsForExistingAPIs_CoversAgents(t *testing.T) {
	metrics.Init()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type: "sqlite", SQLitePath: filepath.Join(t.TempDir(), "agent-sync.db"), GatewayID: "test-gateway",
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	saveTestAgent(t, db, "agent-synced", "agent-cp", "weather-agent")
	saveTestAgent(t, db, "agent-unknown", "", "unknown-agent")
	for _, sub := range []*models.Subscription{
		{ID: "sub-stale", APIID: "agent-synced", SubscriptionToken: "stale-token", Status: models.SubscriptionStatusActive},
		{ID: "sub-kept", APIID: "agent-unknown", SubscriptionToken: "kept-token", Status: models.SubscriptionStatusActive},
	} {
		require.NoError(t, db.SaveSubscription(sub))
	}

	var fetched []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fetched = append(fetched, r.URL.Path)
		switch r.URL.Path {
		case "/apis/agent-cp/subscriptions":
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `[{"id":"sub-cp","apiId":"agent-cp","subscriptionToken":"cp-token","status":"ACTIVE"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := &Client{
		logger: logger, db: db, eventHub: &mockControlPlaneEventHub{}, gatewayID: "test-gateway",
		ctx: context.Background(), state: &ConnectionState{}, stopChan: make(chan struct{}),
		apiUtilsService: utils.NewAPIUtilsService(utils.PlatformAPIConfig{BaseURL: srv.URL, Token: "t"}, srv.Client(), logger),
	}
	client.syncSubscriptionsForExistingAPIs("test-gateway")

	assert.ElementsMatch(t, []string{"/apis/agent-cp/subscriptions", "/apis/agent-unknown/subscriptions"}, fetched)

	synced, err := db.ListSubscriptionsByAPI("agent-synced", "", nil, nil)
	require.NoError(t, err)
	require.Len(t, synced, 1)
	assert.Equal(t, "sub-cp", synced[0].ID)

	kept, err := db.ListSubscriptionsByAPI("agent-unknown", "", nil, nil)
	require.NoError(t, err)
	require.Len(t, kept, 1)
	assert.Equal(t, "sub-kept", kept[0].ID)
}
