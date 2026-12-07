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

package storage

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
)

func newBottomUpTestStore(t *testing.T) *sqlStore {
	t.Helper()
	s := setupTestStorage(t)
	t.Cleanup(func() { _ = s.db.Close() })
	return s
}

func saveGatewayAPI(t *testing.T, s *sqlStore, status models.CPSyncStatus) *models.StoredConfig {
	t.Helper()
	cfg := createTestStoredConfig()
	cfg.Origin = models.OriginGatewayAPI
	cfg.CPSyncStatus = status
	require.NoError(t, s.SaveConfig(cfg))
	return cfg
}

func pendingUUIDs(t *testing.T, s *sqlStore) []string {
	t.Helper()
	apis, err := s.GetPendingBottomUpAPIs()
	require.NoError(t, err)
	var out []string
	for _, a := range apis {
		out = append(out, a.UUID)
	}
	return out
}

func TestGetPendingBottomUpAPIs_SkipsPermanentFailures(t *testing.T) {
	s := newBottomUpTestStore(t)

	pending := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	transient := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	permanent := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	done := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	oldFailure := saveGatewayAPI(t, s, models.CPSyncStatusPending)

	require.NoError(t, s.UpdateCPSyncStatus(transient.UUID, "apim-t", models.CPSyncStatusFailed,
		models.CPSyncInfoData{ID: "apim-t", Error: "503"}.Encode()))
	require.NoError(t, s.UpdateCPSyncStatus(permanent.UUID, "apim-p", models.CPSyncStatusFailed,
		models.CPSyncInfoData{ID: "apim-p", Error: "409", Permanent: true}.Encode()))
	require.NoError(t, s.UpdateCPSyncStatus(done.UUID, "apim-d", models.CPSyncStatusSuccess,
		models.CPSyncInfoData{ID: "apim-d"}.Encode()))
	// A failure written by the previous version: plain text, no JSON, no id.
	require.NoError(t, s.UpdateCPSyncStatus(oldFailure.UUID, "", models.CPSyncStatusFailed, "API import failed with status 409: x"))

	got := pendingUUIDs(t, s)
	assert.ElementsMatch(t, []string{pending.UUID, transient.UUID, oldFailure.UUID}, got,
		"pending, transient failures and old-format failures are retried; permanent failures and successes are not")
}

func TestGetPendingBottomUpAPIs_PermanentFailureReturnsAfterUpdate(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	require.NoError(t, s.UpdateCPSyncStatus(cfg.UUID, "apim-1", models.CPSyncStatusFailed,
		models.CPSyncInfoData{ID: "apim-1", Error: "409", Permanent: true}.Encode()))
	require.Empty(t, pendingUUIDs(t, s), "permanent failure is skipped")

	// A gateway edit (REST update) sets the status back to pending through UpdateConfig.
	loaded, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	loaded.CPSyncStatus = models.CPSyncStatusPending
	require.NoError(t, s.UpdateConfig(loaded))

	assert.Equal(t, []string{cfg.UUID}, pendingUUIDs(t, s), "an updated API is picked up again")
}

func TestUpdateCPSyncStatus_KeepsGivenIDAndInfo(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)

	info := models.CPSyncInfoData{ID: "apim-1", Revision: "rev-1", PreviousID: "apim-0", Error: "boom"}
	require.NoError(t, s.UpdateCPSyncStatus(cfg.UUID, info.ID, models.CPSyncStatusFailed, info.Encode()))

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusFailed, got.CPSyncStatus)
	assert.Equal(t, "apim-1", got.CPArtifactID)
	assert.Equal(t, info, models.ParseCPSyncInfo(got.CPSyncInfo))
}

func TestUpdateConfig_LeavesCPInfoAndArtifactIDUntouched(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)

	// This struct was loaded before the sync finished: it carries no APIM id.
	stale, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	require.Empty(t, stale.CPArtifactID)

	info := models.CPSyncInfoData{ID: "apim-new", Revision: "rev-9"}
	require.NoError(t, s.UpdateCPSyncStatus(cfg.UUID, info.ID, models.CPSyncStatusSuccess, info.Encode()))

	// The REST update then writes the stale struct back with the status set to pending.
	stale.CPSyncStatus = models.CPSyncStatusPending
	stale.CPArtifactID = "apim-OLD" // even a wrong value in the struct must not reach the row
	stale.CPSyncInfo = `{"id":"apim-OLD"}`
	require.NoError(t, s.UpdateConfig(stale))

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, "apim-new", got.CPArtifactID, "UpdateConfig must not overwrite cp_artifact_id")
	assert.Equal(t, info, models.ParseCPSyncInfo(got.CPSyncInfo), "UpdateConfig must not overwrite cp_sync_info")
	assert.Equal(t, models.CPSyncStatusPending, got.CPSyncStatus, "cp_sync_status is still written so an edit marks the API pending")
}

func TestUpdateCPSyncStatusIfUnchanged_WritesStatusWhenNotEdited(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	snapshot, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)

	info := models.CPSyncInfoData{ID: "apim-1", Revision: "rev-1"}
	require.NoError(t, s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, info.ID, models.CPSyncStatusSuccess, info.Encode(), snapshot.UpdatedAt))
	// A second write of the same sync (for example the id stored before the undeploy of the previous version) is still accepted.
	require.NoError(t, s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, info.ID, models.CPSyncStatusSuccess, info.Encode(), snapshot.UpdatedAt))

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusSuccess, got.CPSyncStatus)
	assert.Equal(t, "apim-1", got.CPArtifactID)
	assert.Equal(t, info, models.ParseCPSyncInfo(got.CPSyncInfo))
	assert.True(t, snapshot.UpdatedAt.Equal(got.UpdatedAt), "a sync outcome is not an edit: updated_at must not move")
}

func TestUpdateCPSyncStatusIfUnchanged_KeepsPendingWhenEditedMeanwhile(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	snapshot, err := s.GetConfig(cfg.UUID) // what the sync works on
	require.NoError(t, err)

	// A gateway edit while the sync runs: UpdateConfig sets the status back to pending.
	edited, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	edited.CPSyncStatus = models.CPSyncStatusPending
	require.NoError(t, s.UpdateConfig(edited))

	for _, outcome := range []struct {
		status models.CPSyncStatus
		info   models.CPSyncInfoData
	}{
		{models.CPSyncStatusSuccess, models.CPSyncInfoData{ID: "apim-1", Revision: "rev-1"}},
		{models.CPSyncStatusFailed, models.CPSyncInfoData{ID: "apim-1", Error: "409", Permanent: true}},
	} {
		require.NoError(t, s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, outcome.info.ID, outcome.status, outcome.info.Encode(), snapshot.UpdatedAt))

		got, err := s.GetConfig(cfg.UUID)
		require.NoError(t, err)
		assert.Equal(t, models.CPSyncStatusPending, got.CPSyncStatus, "the edit stays pending, whatever the older content ended with")
		assert.Equal(t, "apim-1", got.CPArtifactID, "the APIM id is kept")
		assert.Equal(t, outcome.info, models.ParseCPSyncInfo(got.CPSyncInfo))
		assert.Equal(t, []string{cfg.UUID}, pendingUUIDs(t, s), "the edited API is picked up by the next pass")
	}
}

func TestUpdateCPSyncStatusIfUnchanged_UnknownUUID(t *testing.T) {
	s := newBottomUpTestStore(t)
	err := s.UpdateCPSyncStatusIfUnchanged("does-not-exist", "", models.CPSyncStatusSuccess, "", time.Now())
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestUpsertConfig_KeepsBottomUpSyncInfoOfGatewayAPIs(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)

	info := models.CPSyncInfoData{ID: "apim-1", Revision: "rev-1", PreviousID: "apim-0"}
	require.NoError(t, s.UpdateCPSyncStatus(cfg.UUID, info.ID, models.CPSyncStatusSuccess, info.Encode()))

	// Re-applying the API (REST update/apply) goes through UpsertConfig with a newer deployed_at.
	reapplied := *cfg
	reapplied.CPSyncStatus = models.CPSyncStatusPending
	reapplied.CPSyncInfo = ""
	reapplied.CPArtifactID = ""
	later := time.Now().Add(time.Minute)
	reapplied.DeployedAt = &later
	affected, err := s.UpsertConfig(&reapplied)
	require.NoError(t, err)
	require.True(t, affected)

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusPending, got.CPSyncStatus, "the API is queued for a new sync")
	assert.Equal(t, "apim-1", got.CPArtifactID)
	assert.Equal(t, info, models.ParseCPSyncInfo(got.CPSyncInfo), "the sync state survives the re-apply")
}

func TestUpsertConfig_ResetsSyncInfoOfControlPlaneAPIs(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := createTestStoredConfig()
	cfg.Origin = models.OriginControlPlane
	cfg.CPSyncStatus = models.CPSyncStatusFailed
	cfg.CPSyncInfo = "old error text"
	require.NoError(t, s.SaveConfig(cfg))

	updated := *cfg
	updated.CPSyncStatus = models.CPSyncStatusSuccess
	updated.CPSyncInfo = ""
	later := time.Now().Add(time.Minute)
	updated.DeployedAt = &later
	affected, err := s.UpsertConfig(&updated)
	require.NoError(t, err)
	require.True(t, affected)

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Empty(t, got.CPSyncInfo, "control-plane artifacts keep the earlier behaviour: sync info is reset on update")
}

func TestGetPendingBottomUpAPIs_UnreadableRowIsAnError(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	_, err := s.db.Exec(`UPDATE rest_apis SET configuration = 'not json' WHERE uuid = ?`, cfg.UUID)
	require.NoError(t, err)

	_, err = s.GetPendingBottomUpAPIs()

	require.Error(t, err)
}

func TestUpdateCPSyncStatusIfUnchanged_DatabaseErrorIsReturned(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	require.NoError(t, s.db.Close())

	err := s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, "apim-1", models.CPSyncStatusSuccess, "{}", cfg.UpdatedAt)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "failed to update cp_sync_status")
}
