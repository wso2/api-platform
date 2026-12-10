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
	"bytes"
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/models"
	"github.com/wso2/api-platform/gateway/gateway-controller/pkg/storage"
)

// defaultSyncBackoff is the production backoff, captured before any test replaces it.
var defaultSyncBackoff = syncRetryBackoff

func TestSyncRetryBackoff_GrowsWithTheAttempt(t *testing.T) {
	assert.Equal(t, 2*time.Second, defaultSyncBackoff(1))
	assert.Equal(t, 4*time.Second, defaultSyncBackoff(2))
}

// faultyDB makes the sync's database calls fail.
type faultyDB struct {
	storage.Storage
	pendingErr error
	writeErr   error
	// pendingWriteErr fails only the writes that store a pending status.
	pendingWriteErr error
	// beforeStatusWrite runs just before a conditional status write reaches the database, so a
	// test can land an edit inside the window the compare-and-set has to protect.
	beforeStatusWrite func(uuid string, status models.CPSyncStatus)
}

func (d *faultyDB) GetPendingBottomUpAPIs() ([]*models.StoredConfig, error) {
	if d.pendingErr != nil {
		return nil, d.pendingErr
	}
	return d.Storage.GetPendingBottomUpAPIs()
}

func (d *faultyDB) UpdateCPSyncStatus(uuid, cpArtifactID string, status models.CPSyncStatus, reason string) error {
	if d.writeErr != nil {
		return d.writeErr
	}
	if d.pendingWriteErr != nil && status == models.CPSyncStatusPending {
		return d.pendingWriteErr
	}
	return d.Storage.UpdateCPSyncStatus(uuid, cpArtifactID, status, reason)
}

func (d *faultyDB) UpdateCPSyncStatusIfUnchanged(uuid, cpArtifactID string, status models.CPSyncStatus, reason string, expectedUpdatedAt time.Time) (time.Time, bool, error) {
	if d.writeErr != nil {
		return time.Time{}, false, d.writeErr
	}
	if d.pendingWriteErr != nil && status == models.CPSyncStatusPending {
		return time.Time{}, false, d.pendingWriteErr
	}
	if d.beforeStatusWrite != nil {
		d.beforeStatusWrite(uuid, status)
	}
	return d.Storage.UpdateCPSyncStatusIfUnchanged(uuid, cpArtifactID, status, reason, expectedUpdatedAt)
}

func TestSync_NoDatabaseIsAnError(t *testing.T) {
	c, _ := newSyncTestClient(t)
	c.db = nil
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(newFakeAPIM(t).config()))
}

func TestSync_PendingQueryFailureIsReturned(t *testing.T) {
	c, _ := newSyncTestClient(t)
	c.db = &faultyDB{Storage: c.db, pendingErr: errors.New("database unavailable")}
	assert.Error(t, c.SyncArtifactsToOnPremAPIM(newFakeAPIM(t).config()))
}

func TestSync_FailedStatusWriteIsLoggedAndDoesNotStopTheRun(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	var logs bytes.Buffer
	c.logger = slog.New(slog.NewTextHandler(&logs, nil))
	c.db = &faultyDB{Storage: c.db, writeErr: errors.New("database unavailable")}
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	assert.Equal(t, 1, f.count("import"), "the import still ran")
	assert.Contains(t, logs.String(), "failed to record sync status")
	assert.Equal(t, models.CPSyncStatusPending, readSyncRow(t, db, uuid).Status, "the row stays pending and is picked up again")
}

func TestSync_ImportResponseWithoutAnIDIsATransientFailure(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	f.emptyImportID = true
	uuid := seedGatewayAPI(t, db, shopV("v2"))

	runSync(t, c, f)

	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Contains(t, row.Info.Error, "did not contain an API id")
	assert.Empty(t, row.Info.ID, "no id is invented")
}

// The previous id must be stored before the old version is undeployed: if it cannot be, the old
// version is left deployed and the next sync finishes the job.
func TestSync_FailedCheckpointWriteLeavesThePreviousVersionDeployed(t *testing.T) {
	c, db := newSyncTestClient(t)
	f := newFakeAPIM(t)
	uuid := syncedShop(t, c, f)
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	c.db = &faultyDB{Storage: c.db, pendingWriteErr: errors.New("database unavailable")}

	runSync(t, c, f)

	assert.Equal(t, 0, f.count("undeploy"), "the old version is not touched without a stored previous id")
	assert.True(t, f.get("apim-1").Deployed)
	row := readSyncRow(t, db, uuid)
	assert.Equal(t, models.CPSyncStatusFailed, row.Status)
	assert.False(t, row.Info.Permanent)
	assert.Equal(t, "apim-2", row.Info.ID)
	assert.Equal(t, "apim-1", row.Info.PreviousID)

	c.db = db
	editGatewayAPI(t, db, uuid, shopV("v3"), models.StateDeployed)
	runSync(t, c, f)
	assert.Equal(t, models.CPSyncStatusSuccess, readSyncRow(t, db, uuid).Status)
	assert.False(t, f.get("apim-1").Deployed)
}
