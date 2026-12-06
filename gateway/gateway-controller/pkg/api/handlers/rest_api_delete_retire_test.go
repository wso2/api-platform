/*
 * Copyright (c) 2025, WSO2 LLC. (https://www.wso2.com).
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

package handlers

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/service/restapi"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// onPremControlPlane is an on-prem control plane whose APIM sync is a test hook.
type onPremControlPlane struct {
	*MockControlPlaneClient
	sync func() error
}

func (c *onPremControlPlane) IsOnPrem() bool { return true }

func (c *onPremControlPlane) SyncArtifactsToOnPremAPIM(*utils.APIMConfig) error {
	if c.sync == nil {
		return nil
	}
	return c.sync()
}

const pendingRetireInfo = `{"id":"apim-1","revision":"rev-1","previousId":"apim-0","previousRevision":"rev-0"}`

// newDeleteRetireServer builds a server whose REST API service talks to cp, and seeds a
// gateway-originated API that was synced to APIM with the given sync info.
func newDeleteRetireServer(t *testing.T, cp *onPremControlPlane, syncInfo string) (*APIServer, *MockStorage, *mockEventHub, *models.StoredConfig) {
	t.Helper()
	server := createTestAPIServer()
	db := server.db.(*MockStorage)
	hub := &mockEventHub{}
	attachTestEventHub(server, hub, "test-gateway")
	server.restAPIService = restapi.NewRestAPIService(
		server.store, server.db, nil, nil,
		server.deploymentService, server.apiKeyXDSManager, cp,
		server.routerConfig, server.systemConfig,
		server.httpClient, server.parser, server.validator, server.logger, hub, nil,
	)
	server.RestAPIHandler = NewRestAPIHandler(server.restAPIService, server.logger)

	cfg := createTestStoredConfig("0000-test-id-0000-000000000001", "test-api", "v2", "/test")
	cfg.Handle = "test-handle"
	cfg.Origin = models.OriginGatewayAPI
	cfg.CPSyncStatus = models.CPSyncStatusSuccess
	cfg.CPArtifactID = "apim-1"
	cfg.CPSyncInfo = syncInfo
	require.NoError(t, db.SaveConfig(cfg))
	db.apiKeys["key-1"] = &models.APIKey{UUID: "key-1", APIKey: "secret", ArtifactUUID: cfg.UUID, Name: "default", Status: models.APIKeyStatusActive}
	return server, db, hub, cfg
}

func deleteHandle(server *APIServer) int {
	w, r := createTestContext("DELETE", "/rest-apis/test-handle", nil)
	server.DeleteRestAPI(w, r, "test-handle")
	return w.Code
}

func newOnPremCP(syncFn func() error) *onPremControlPlane {
	return &onPremControlPlane{MockControlPlaneClient: &MockControlPlaneClient{}, sync: syncFn}
}

// A retire that is still pending after the undeploy attempt must keep the row, the API keys and
// send no DELETE event: the row is the only record of the previous APIM version.
func TestDeleteRestAPI_KeepsRowWhileRetireIsPending(t *testing.T) {
	cp := newOnPremCP(func() error { return errors.New("APIM 400 on retire") })
	server, db, hub, cfg := newDeleteRetireServer(t, cp, pendingRetireInfo)

	assert.Equal(t, http.StatusConflict, deleteHandle(server))

	kept, err := db.GetConfig(cfg.UUID)
	require.NoError(t, err, "the row must be kept")
	assert.Equal(t, "apim-0", models.ParseCPSyncInfo(kept.CPSyncInfo).PreviousID, "the checkpoint must survive")
	assert.Equal(t, models.StateUndeployed, kept.DesiredState)
	assert.NotEmpty(t, db.apiKeys)
	assert.Empty(t, hub.publishedEvents)
}

// Once the undeploy sync has retired the previous version (checkpoint cleared) the delete goes through.
func TestDeleteRestAPI_DeletesAfterRetireCompletes(t *testing.T) {
	var db *MockStorage
	var uuid string
	cp := newOnPremCP(func() error {
		return db.UpdateCPSyncStatus(uuid, "", models.CPSyncStatusSuccess, `{"id":"apim-1","revision":"rev-1"}`)
	})
	server, d, hub, cfg := newDeleteRetireServer(t, cp, pendingRetireInfo)
	db, uuid = d, cfg.UUID

	assert.Equal(t, http.StatusOK, deleteHandle(server))

	_, err := db.GetConfig(cfg.UUID)
	require.Error(t, err)
	assert.Empty(t, db.apiKeys)
	require.Len(t, hub.publishedEvents, 1)
}

// With no checkpoint the delete keeps its earlier behaviour: an undeploy failure is only logged.
func TestDeleteRestAPI_UndeployFailureWithoutCheckpointStillDeletes(t *testing.T) {
	cp := newOnPremCP(func() error { return errors.New("APIM unreachable") })
	server, db, _, cfg := newDeleteRetireServer(t, cp, `{"id":"apim-1","revision":"rev-1"}`)

	assert.Equal(t, http.StatusOK, deleteHandle(server))

	_, err := db.GetConfig(cfg.UUID)
	require.Error(t, err)
}

// If the row cannot be marked for undeploy, a pending checkpoint still blocks the delete,
// while a row without one is deleted as before.
func TestDeleteRestAPI_MarkFailureBlocksOnlyWhenRetireIsPending(t *testing.T) {
	t.Run("checkpoint pending", func(t *testing.T) {
		cp := newOnPremCP(nil)
		server, db, hub, cfg := newDeleteRetireServer(t, cp, pendingRetireInfo)
		db.updateErr = errors.New("db write failed")

		assert.Equal(t, http.StatusConflict, deleteHandle(server))

		_, err := db.GetConfig(cfg.UUID)
		require.NoError(t, err)
		assert.Empty(t, hub.publishedEvents)
	})
	t.Run("no checkpoint", func(t *testing.T) {
		cp := newOnPremCP(nil)
		server, db, _, cfg := newDeleteRetireServer(t, cp, `{"id":"apim-1","revision":"rev-1"}`)
		db.updateErr = errors.New("db write failed")

		assert.Equal(t, http.StatusOK, deleteHandle(server))

		_, err := db.GetConfig(cfg.UUID)
		require.Error(t, err)
	})
}

// If the row cannot be read back after the sync, the retire state is unknown, so the row stays.
func TestDeleteRestAPI_UnreadableRowAfterSyncKeepsRow(t *testing.T) {
	var db *MockStorage
	cp := newOnPremCP(func() error { db.getErr = errors.New("db read failed"); return nil })
	server, d, hub, _ := newDeleteRetireServer(t, cp, pendingRetireInfo)
	db = d

	assert.Equal(t, http.StatusConflict, deleteHandle(server))
	assert.Empty(t, hub.publishedEvents)
}
