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

package restapi

import (
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	api "github.com/wso2/api-platform/gateway/gateway-controller/pkg/api/management"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/controlplane"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/metrics"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/utils"
)

// undeployRecorder stands in for the control plane client; only the calls the delete makes are real.
type undeployRecorder struct {
	controlplane.ControlPlaneClient
	finished bool
	calls    int
	api      *models.StoredConfig
	wait     time.Duration
}

func (u *undeployRecorder) IsOnPrem() bool { return true }
func (u *undeployRecorder) GetAPIMConfig() *utils.APIMConfig {
	return &utils.APIMConfig{Host: "apim.example.com"}
}
func (u *undeployRecorder) UndeployFromOnPremAPIM(_ *utils.APIMConfig, a *models.StoredConfig, wait time.Duration) bool {
	u.calls++
	u.api, u.wait = a, wait
	return u.finished
}

func newDeleteTestService(t *testing.T, cp controlplane.ControlPlaneClient) (*RestAPIService, storage.Storage) {
	t.Helper()
	metrics.Init()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	db, err := storage.NewStorage(storage.BackendConfig{
		Type:       "sqlite",
		SQLitePath: filepath.Join(t.TempDir(), "delete.db"),
		GatewayID:  "test-gateway",
	}, logger)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return &RestAPIService{db: db, controlPlaneClient: cp, logger: logger}, db
}

func saveSyncedGatewayAPI(t *testing.T, db storage.Storage) *models.StoredConfig {
	t.Helper()
	cfg := api.RestAPI{
		ApiVersion: api.RestAPIApiVersionGatewayApiPlatformWso2Comv1,
		Kind:       api.RestAPIKindRestApi,
		Metadata:   api.Metadata{Name: "shop"},
		Spec:       api.APIConfigData{DisplayName: "Shop", Version: "v1", Context: "/shop"},
	}
	info := models.CPSyncInfoData{ID: "apim-1", Revision: "rev-1"}
	stored := &models.StoredConfig{
		UUID: "uuid-shop", Kind: models.KindRestApi, Handle: "shop", DisplayName: "Shop", Version: "v1",
		Configuration: cfg, SourceConfiguration: cfg, DesiredState: models.StateDeployed,
		Origin: models.OriginGatewayAPI, CPSyncStatus: models.CPSyncStatusSuccess, CPSyncInfo: info.Encode(),
		CPArtifactID: "apim-1", CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	require.NoError(t, db.SaveConfig(stored))
	return stored
}

func TestUndeployBeforeDelete_PassesAFreshCopyMarkedUndeployedAndBoundsTheWait(t *testing.T) {
	rec := &undeployRecorder{finished: true}
	s, db := newDeleteTestService(t, rec)
	stored := saveSyncedGatewayAPI(t, db)

	s.undeployFromAPIMBeforeDelete(stored, s.logger)

	require.Equal(t, 1, rec.calls)
	assert.Equal(t, apimUndeployWaitOnDelete, rec.wait)
	assert.Less(t, rec.wait, 60*time.Second, "the wait must stay below the default write timeout")
	assert.Equal(t, models.StateUndeployed, rec.api.DesiredState)
	assert.Equal(t, models.CPSyncStatusPending, rec.api.CPSyncStatus)
	assert.Equal(t, "apim-1", models.ParseCPSyncInfo(rec.api.CPSyncInfo).ID, "the APIM id is kept for the undeploy")
	row, err := db.GetConfig(stored.UUID)
	require.NoError(t, err)
	assert.True(t, rec.api.UpdatedAt.Equal(row.UpdatedAt), "the copy is the row as stored, so its status write is not seen as an edit")
}

func TestUndeployBeforeDelete_ASlowUndeployDoesNotStopTheDelete(t *testing.T) {
	rec := &undeployRecorder{finished: false}
	s, db := newDeleteTestService(t, rec)
	stored := saveSyncedGatewayAPI(t, db)

	s.undeployFromAPIMBeforeDelete(stored, s.logger) // must return, not hang or fail

	require.NoError(t, db.DeleteConfig(stored.UUID))
	_, err := db.GetConfig(stored.UUID)
	assert.True(t, storage.IsNotFoundError(err))
	assert.Equal(t, 1, rec.calls)
}

func TestUndeployBeforeDelete_SkipsWhatWasNeverSyncedOrIsNotFromTheGateway(t *testing.T) {
	rec := &undeployRecorder{finished: true}
	s, db := newDeleteTestService(t, rec)
	stored := saveSyncedGatewayAPI(t, db)

	neverSynced := *stored
	neverSynced.CPSyncInfo = ""
	s.undeployFromAPIMBeforeDelete(&neverSynced, s.logger)
	fromAPIM := *stored
	fromAPIM.Origin = models.OriginControlPlane
	s.undeployFromAPIMBeforeDelete(&fromAPIM, s.logger)

	assert.Equal(t, 0, rec.calls)
}
