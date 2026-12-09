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

func TestGetPendingBottomUpAPIs_UnreadableRowIsAnError(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	_, err := s.db.Exec(`UPDATE rest_apis SET configuration = 'not json' WHERE uuid = ?`, cfg.UUID)
	require.NoError(t, err)

	_, err = s.GetPendingBottomUpAPIs()

	require.Error(t, err)
}

// An edit that reaches the store through UpsertConfig carries no cp_sync_info. The stored
// record (APIM id, revision, a previous version still to be undeployed) must survive it, and
// the API must be picked up again.
func TestUpsertConfig_UpdateKeepsTheStoredSyncInfo(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	info := models.CPSyncInfoData{ID: "apim-2", Revision: "rev-1", PreviousID: "apim-1", PreviousRevision: "rev-0", Error: "boom", Permanent: true}
	require.NoError(t, s.UpdateCPSyncStatus(cfg.UUID, info.ID, models.CPSyncStatusFailed, info.Encode()))
	require.Empty(t, pendingUUIDs(t, s))

	edit := createTestStoredConfig()
	edit.UUID = cfg.UUID
	edit.Handle = cfg.Handle
	edit.Origin = models.OriginGatewayAPI
	edit.CPSyncStatus = models.CPSyncStatusPending
	deployedAt := time.Now().Add(time.Hour)
	edit.DeployedAt = &deployedAt
	applied, err := s.UpsertConfig(edit)
	require.NoError(t, err)
	require.True(t, applied)

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusPending, got.CPSyncStatus)
	assert.Equal(t, info, models.ParseCPSyncInfo(got.CPSyncInfo), "the previous version is not forgotten")
	assert.Equal(t, []string{cfg.UUID}, pendingUUIDs(t, s), "the edited API is picked up again")
}

// When the incoming config does carry sync info, it is stored as given.
func TestUpsertConfig_UpdateStoresGivenSyncInfo(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)

	edit := createTestStoredConfig()
	edit.UUID = cfg.UUID
	edit.Handle = cfg.Handle
	edit.Origin = models.OriginGatewayAPI
	edit.CPSyncStatus = models.CPSyncStatusPending
	edit.CPSyncInfo = models.CPSyncInfoData{ID: "apim-9"}.Encode()
	deployedAt := time.Now().Add(time.Hour)
	edit.DeployedAt = &deployedAt
	_, err := s.UpsertConfig(edit)
	require.NoError(t, err)

	got, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, "apim-9", models.ParseCPSyncInfo(got.CPSyncInfo).ID)
}

func TestUpdateCPSyncStatusIfUnchanged_WritesWhenNobodyEdited(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	loaded, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)

	at, applied, err := s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, "apim-1", models.CPSyncStatusSuccess,
		models.CPSyncInfoData{ID: "apim-1"}.Encode(), loaded.UpdatedAt)
	require.NoError(t, err)
	require.True(t, applied)

	after, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusSuccess, after.CPSyncStatus)
	assert.Equal(t, "apim-1", after.CPArtifactID)
	assert.True(t, after.UpdatedAt.Equal(at), "the returned updated_at is exactly what was stored")

	// The returned value works as the expected value of the next conditional write.
	_, applied, err = s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, "apim-1", models.CPSyncStatusSuccess,
		models.CPSyncInfoData{ID: "apim-1"}.Encode(), at)
	require.NoError(t, err)
	assert.True(t, applied, "a chain of own writes is not mistaken for an edit")
}

func TestUpdateCPSyncStatusIfUnchanged_LeavesAnEditedRowUntouched(t *testing.T) {
	s := newBottomUpTestStore(t)
	cfg := saveGatewayAPI(t, s, models.CPSyncStatusPending)
	loaded, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)

	// A gateway edit lands after the caller read the row.
	time.Sleep(2 * time.Millisecond)
	edited, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	edited.CPSyncStatus = models.CPSyncStatusPending
	require.NoError(t, s.UpdateConfig(edited))

	_, applied, err := s.UpdateCPSyncStatusIfUnchanged(cfg.UUID, "apim-1", models.CPSyncStatusSuccess,
		models.CPSyncInfoData{ID: "apim-1"}.Encode(), loaded.UpdatedAt)
	require.NoError(t, err)
	assert.False(t, applied)

	after, err := s.GetConfig(cfg.UUID)
	require.NoError(t, err)
	assert.Equal(t, models.CPSyncStatusPending, after.CPSyncStatus, "the edit's pending status survives")
	assert.Empty(t, after.CPArtifactID)
}

func TestUpdateCPSyncStatusIfUnchanged_UnknownRowIsNotApplied(t *testing.T) {
	s := newBottomUpTestStore(t)
	_, applied, err := s.UpdateCPSyncStatusIfUnchanged("no-such-uuid", "x", models.CPSyncStatusSuccess, "", time.Now())
	require.NoError(t, err)
	assert.False(t, applied)
}
